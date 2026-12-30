package skipdetect

import (
	"os"
	"syscall"
)

func signatureIdentity(info os.FileInfo) fileRevision {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileRevision{}
	}
	return fileRevision{
		device:  uint64(uint32(stat.Dev)), // #nosec G115 -- raw device bits, compared only for equality.
		inode:   uint64(stat.Ino),
		changed: stat.Ctimespec.Nano(),
	}
}
