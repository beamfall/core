//go:build linux

package store

import (
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// folderBirth returns when the folder at path was made, or "" when its file
// system does not keep that date.
func folderBirth(path string) string {
	if fs, err := filesystemAt(path); err != nil || !fs.keepsCreationDate() {
		return ""
	}
	var stat unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BTIME, &stat); err != nil || stat.Mask&unix.STATX_BTIME == 0 {
		return ""
	}
	return strconv.FormatInt(time.Unix(stat.Btime.Sec, int64(stat.Btime.Nsec)).UnixNano(), 10)
}
