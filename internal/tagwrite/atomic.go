package tagwrite

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"time"
)

// ErrConcurrentModification is returned when the target file's identity
// (size, mtime, inode) changed between pre-read and atomic rename (TOCTOU).
var ErrConcurrentModification = errors.New("tagwrite: target file changed before atomic swap")

// FileIdentity captures the stat identity used for TOCTOU verification.
type FileIdentity struct {
	Size    int64
	ModTime time.Time
	Inode   uint64
	Dev     uint64
	Mode    fs.FileMode
}

// StatIdentity reads the current FileIdentity of rel inside root using Lstat
// and refuses symlinks and non-regular files.
func StatIdentity(root *os.Root, rel string) (FileIdentity, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return FileIdentity{}, err
	}
	if !info.Mode().IsRegular() {
		return FileIdentity{}, fmt.Errorf("%w: target %q is not a regular file", ErrMutationRefused, rel)
	}
	return fileIdentityFromInfo(info), nil
}

func fileIdentityMatches(a, b FileIdentity) bool {
	if a.Size != b.Size {
		return false
	}
	if !a.ModTime.Equal(b.ModTime) {
		return false
	}
	if a.Inode != 0 && b.Inode != 0 && (a.Inode != b.Inode || a.Dev != b.Dev) {
		return false
	}
	return true
}

func randomTempName(base string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf(".%s.beamfall-tmp-%s", base, hex.EncodeToString(buf[:])), nil
}

// AtomicWriteFile writes data to a sibling temp file inside root (O_CREATE|O_EXCL),
// fsyncs it, preserves the original owner, group, mode, extended attributes and access
// rules as far as the system allows (and optionally mtime), verifies expected
// identity (size, mtime, inode) to prevent TOCTOU races, renames into place, and
// fsyncs the parent directory. A new file gets the mode that the folder and the umask
// give any new file.
func AtomicWriteFile(root *os.Root, rel string, data []byte, expected *FileIdentity, opts WriteOptions) (fs.FileInfo, error) {
	return AtomicWriteFunc(root, rel, expected, opts, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// AtomicWriteFunc streams content into a sibling temp file inside root via writeFn,
// then performs the full fsync + attribute/timestamp preservation + TOCTOU check + rename + syncDir.
func AtomicWriteFunc(root *os.Root, rel string, expected *FileIdentity, opts WriteOptions, writeFn func(f *os.File) error) (fs.FileInfo, error) {
	if root == nil {
		return nil, errors.New("tagwrite: nil os.Root")
	}
	clean := path.Clean(rel)
	dir := path.Dir(clean)
	base := path.Base(clean)

	tmpName, err := randomTempName(base)
	if err != nil {
		return nil, fmt.Errorf("tagwrite: generate temp name: %w", err)
	}
	tmpRel := tmpName
	if dir != "." && dir != "" {
		tmpRel = path.Join(dir, tmpName)
	}

	perm := fs.FileMode(0o600) // until the original's mode is known to fit
	if expected == nil {
		perm = 0o666
	}
	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
	if err != nil {
		return nil, fmt.Errorf("tagwrite: create sibling temp: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpRel)
		}
	}()

	if expected != nil {
		dropAccessRules(f)
	}
	if err := writeFn(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	keepTimes := opts.PreserveTimestamps && expected != nil && !expected.ModTime.IsZero()
	if expected != nil {
		original, info, err := openExpected(root, clean, *expected)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		keepFileMeta(original, info, f, func() {
			// A new owner or new rules can stop a change of the times below.
			if keepTimes {
				_ = root.Chtimes(tmpRel, expected.ModTime, expected.ModTime)
			}
		})
		if original != nil {
			_ = original.Close()
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("tagwrite: fsync temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("tagwrite: close temp: %w", err)
	}

	if keepTimes {
		// Closing the file can change its times on Windows.
		info, err := root.Lstat(tmpRel)
		if err == nil && !info.ModTime().Equal(expected.ModTime) {
			err = root.Chtimes(tmpRel, expected.ModTime, expected.ModTime)
		}
		if err != nil {
			return nil, fmt.Errorf("tagwrite: preserve timestamps: %w", err)
		}
	}

	// TOCTOU check right before rename.
	if expected != nil {
		cur, err := StatIdentity(root, clean)
		if err != nil {
			return nil, fmt.Errorf("%w: re-stat failed: %v", ErrConcurrentModification, err)
		}
		if !fileIdentityMatches(*expected, cur) {
			return nil, fmt.Errorf("%w: size=%d->%d mtime=%v->%v inode=%d->%d",
				ErrConcurrentModification,
				expected.Size, cur.Size,
				expected.ModTime, cur.ModTime,
				expected.Inode, cur.Inode,
			)
		}
	}

	if opts.Journal != nil {
		if err := opts.Journal.replace(root, clean, tmpRel, expected); err != nil {
			return nil, err
		}
	} else if err := root.Rename(tmpRel, clean); err != nil {
		return nil, fmt.Errorf("tagwrite: atomic rename: %w", err)
	}
	cleanup = false

	if err := syncDir(root, dir); err != nil {
		return nil, fmt.Errorf("tagwrite: sync parent dir: %w", err)
	}
	return root.Stat(clean)
}

// openExpected opens the file if it is the expected one. The file is nil when it
// cannot be opened, for the caller has its content already.
func openExpected(root *os.Root, name string, expected FileIdentity) (*os.File, fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || !fileIdentityMatches(expected, fileIdentityFromInfo(info)) {
		return nil, nil, fmt.Errorf("%w: %q", errors.Join(ErrConcurrentModification, err), name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, info, nil
	}
	is, err := f.Stat()
	if err != nil || !os.SameFile(info, is) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: %q", errors.Join(ErrConcurrentModification, err), name)
	}
	return f, is, nil
}

// syncDir opens the parent directory inside root and fsyncs it so the rename is durable.
func syncDir(root *os.Root, dirRel string) error {
	if dirRel == "" {
		dirRel = "."
	}
	d, err := root.Open(dirRel)
	if err != nil {
		return err
	}
	err = d.Sync()
	closeErr := d.Close()
	if err != nil {
		// Some filesystems (e.g. tmpfs or Windows) return EINVAL/EBADF on dir fsync.
		if isBenignDirSyncErr(err) {
			return closeErr
		}
		return err
	}
	return closeErr
}
