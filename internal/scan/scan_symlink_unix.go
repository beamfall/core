//go:build unix

package scan

import (
	"io/fs"
	"syscall"
)

func identityOf(info fs.FileInfo) (dirIdentity, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return dirIdentity{}, false
	}
	return dirIdentity{dev: uint64(stat.Dev), ino: uint64(stat.Ino)}, true //nolint:unconvert,gosec // Dev and Ino widths and signedness differ by platform; the value is only compared.
}
