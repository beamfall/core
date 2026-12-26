//go:build linux

package store

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

const zfsSuperMagic = 0x2fc12fc1

// FilesystemID names the filesystem dir is on: its type, then ":" and its own
// ID on the filesystems that derive that ID from the disk (ext2/3/4, Btrfs and
// ZFS). The rest report zero (NFS, FUSE) or the device number (XFS, FAT), which
// identifies nothing across a remount, so they are named by type alone.
func FilesystemID(dir string) (string, error) {
	var stat unix.Statfs_t
	err := unix.Statfs(dir, &stat)
	for errors.Is(err, unix.EINTR) {
		err = unix.Statfs(dir, &stat)
	}
	if err != nil {
		return "", err
	}
	kind := uint32(stat.Type) // #nosec G115 -- filesystem magics are 32-bit; some platforms sign-extend them.
	switch kind {
	case unix.EXT4_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, zfsSuperMagic:
		return fmt.Sprintf("%x:%08x%08x", kind, uint32(stat.Fsid.Val[0]), uint32(stat.Fsid.Val[1])), nil // #nosec G115 -- raw ID bits.
	}
	return fmt.Sprintf("%x", kind), nil
}
