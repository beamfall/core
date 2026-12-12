//go:build unix

package app

import (
	"os"
	"syscall"
)

// sameDevice reports whether two files live on one device; ok is false when
// the platform data is unavailable.
func sameDevice(a, b os.FileInfo) (same, ok bool) {
	aStat, aOK := a.Sys().(*syscall.Stat_t)
	bStat, bOK := b.Sys().(*syscall.Stat_t)
	if !aOK || !bOK {
		return false, false
	}
	return aStat.Dev == bStat.Dev, true
}
