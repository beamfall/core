//go:build darwin

package store

import (
	"os"
	"strconv"
	"syscall"
	"time"
)

// folderBirth returns when the folder at path was made, or "" when the file
// system does not say.
func folderBirth(path string) string {
	info, err := os.Stat(path) //nolint:gosec // a mount point, found by the caller or journaled by the batch.
	if err != nil {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return strconv.FormatInt(time.Unix(stat.Birthtimespec.Unix()).UnixNano(), 10)
}
