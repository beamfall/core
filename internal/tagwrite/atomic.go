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
	// Links is how many names the file has, 0 where that is not known.
	Links uint64
	Mode  fs.FileMode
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

// checkLinks refuses a file that has other names. A replacement would leave those
// with the old content, and the volume with two copies.
func (id FileIdentity) checkLinks() error {
	if id.Links > 1 {
		return fmt.Errorf("%w: the file has %d hard links", ErrMutationRefused, id.Links)
	}
	return nil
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

// AtomicWriteFile writes data to a sibling temp file inside root (O_CREATE|O_EXCL, 0600),
// fsyncs it, preserves the original owner, mode, extended attributes and access rules
// (and optionally mtime), verifies expected
// identity (size, mtime, inode) to prevent TOCTOU races, renames into place, and
// fsyncs the parent directory.
func AtomicWriteFile(root *os.Root, rel string, data []byte, expected *FileIdentity, opts WriteOptions) (fs.FileInfo, error) {
	return AtomicWriteFunc(root, rel, expected, opts, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// AtomicWriteFunc streams content into a sibling temp file inside root via writeFn,
// then performs the full fsync + mode/timestamp preservation + TOCTOU check + rename + syncDir.
func AtomicWriteFunc(root *os.Root, rel string, expected *FileIdentity, opts WriteOptions, writeFn func(f *os.File) error) (fs.FileInfo, error) {
	if root == nil {
		return nil, errors.New("tagwrite: nil os.Root")
	}
	if expected != nil {
		if err := expected.checkLinks(); err != nil {
			return nil, err
		}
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

	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("tagwrite: create sibling temp: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpRel)
		}
	}()

	// The attributes come first, so that a file whose attributes cannot be kept
	// is refused before the work.
	var original *os.File
	var meta fileMeta
	if expected != nil {
		original, err = openExpected(root, clean, *expected)
		if err == nil {
			defer original.Close()
			meta, err = copyFileMeta(original, f)
		}
		if err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	if err := writeFn(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	if original != nil {
		if err := checkFileMeta(meta, original, f); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("tagwrite: fsync temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("tagwrite: close temp: %w", err)
	}

	if opts.PreserveTimestamps && expected != nil && !expected.ModTime.IsZero() {
		if err := root.Chtimes(tmpRel, expected.ModTime, expected.ModTime); err != nil {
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

// checkReplaceable refuses a file that AtomicWriteFunc would refuse whatever the
// new content is.
func checkReplaceable(root *os.Root, name string, expected FileIdentity) error {
	errChecked := errors.New("checked")
	_, err := AtomicWriteFunc(root, name, &expected, WriteOptions{}, func(*os.File) error { return errChecked })
	if errors.Is(err, errChecked) {
		return nil
	}
	return err
}

// openExpected opens the file if it is the expected one.
func openExpected(root *os.Root, name string, expected FileIdentity) (*os.File, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%w: open: %w", ErrConcurrentModification, err)
	}
	info, err := f.Stat()
	if err == nil && !fileIdentityMatches(expected, fileIdentityFromInfo(info)) {
		err = ErrConcurrentModification
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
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
