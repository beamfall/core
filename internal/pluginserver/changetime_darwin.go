package pluginserver

import (
	"os"
	"syscall"
	"time"
)

// fileChangeTime returns the inode change time, which the kernel sets on every
// write, rename and timestamp change and no caller can choose.
func fileChangeTime(info os.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Ctimespec.Unix()), true
}
