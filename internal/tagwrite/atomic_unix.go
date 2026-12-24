//go:build unix

package tagwrite

import (
	"errors"
	"io/fs"
	"syscall"
)

func fileIdentityFromInfo(info fs.FileInfo) FileIdentity {
	id := FileIdentity{
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    info.Mode(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		id.Inode = st.Ino
		id.Dev = uint64(st.Dev) //nolint:gosec // G115: device IDs are opaque identifiers.
		id.Links = uint64(st.Nlink)
	}
	return id
}

func fileOwner(info fs.FileInfo) (uid, gid uint32) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return st.Uid, st.Gid
	}
	return 0, 0
}

func isBenignDirSyncErr(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.ENOTSUP)
}
