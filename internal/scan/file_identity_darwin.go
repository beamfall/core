//go:build darwin

package scan

import (
	"io/fs"
	"syscall"

	"github.com/beamfall/core/internal/store"
)

// fileIdentityOf reads the device, inode and ctime a scan keys change
// detection on (CORE-0701); a zero identity when the stat carries no inode.
func fileIdentityOf(info fs.FileInfo) store.FileIdentity {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return store.FileIdentity{}
	}
	return store.FileIdentity{
		Device:  int64(uint32(stat.Dev)), // #nosec G115 -- raw dev_t bits, compared for equality only.
		Inode:   int64(stat.Ino),         // #nosec G115 -- raw inode bits, compared for equality only.
		CtimeNS: stat.Ctimespec.Nano(),
	}
}
