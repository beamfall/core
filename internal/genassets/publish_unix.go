//go:build unix

package genassets

import (
	"io/fs"
	"syscall"
)

type fileID struct {
	dev uint64
	ino uint64
}

func fileIdentity(info fs.FileInfo) (fileID, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return fileID{}, false
	}
	// #nosec G115 -- device numbers are opaque equality keys; sign extension on Darwin is injective.
	return fileID{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}
