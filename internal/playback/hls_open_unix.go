//go:build unix

package playback

import (
	"fmt"
	"io/fs"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// openChecked opens dir/name relative to the root without following a final
// symlink (os.Root.OpenFile ignores O_NOFOLLOW) and without blocking on a
// FIFO. It accepts only a regular file with one link. A file unlinked between
// open and fstat reads as fs.ErrNotExist, so the caller can retry the name.
func (p *stagePublisher) openChecked(dir, name string) (*os.File, error) {
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		return nil, &os.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	d, err := p.root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	raw, err := d.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var openErr error
	if err := raw.Control(func(dirfd uintptr) {
		fd, openErr = unix.Openat(int(dirfd), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) // #nosec G115 -- a kernel file descriptor fits in an int
	}); err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: openErr}
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	switch {
	case err != nil:
	case uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG:
		err = fmt.Errorf("%w: %s is not a regular file", errStagedOutput, name)
	case st.Nlink == 0:
		err = &os.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	case st.Nlink != 1:
		err = fmt.Errorf("%w: %s has %d links", errStagedOutput, name, st.Nlink)
	default:
		err = unix.SetNonblock(fd, false)
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
