//go:build !unix

package tagwrite

import "io/fs"

func fileIdentityFromInfo(info fs.FileInfo) FileIdentity {
	return FileIdentity{
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    info.Mode(),
	}
}

func fileOwner(fs.FileInfo) (uid, gid uint32) { return 0, 0 }

func isBenignDirSyncErr(error) bool {
	return true
}
