//go:build unix

package encderiv

import (
	"os"
	"syscall"
)

// ownerUID reports the user that owns the file info describes.
func ownerUID(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
