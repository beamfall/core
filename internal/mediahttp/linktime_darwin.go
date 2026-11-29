package mediahttp

import (
	"io/fs"
	"syscall"
	"time"
)

// linkChangedAt reports when a link last changed: its inode change time, which
// creating, renaming or retargeting it all advance.
func linkChangedAt(info fs.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Ctimespec.Unix()), true
}
