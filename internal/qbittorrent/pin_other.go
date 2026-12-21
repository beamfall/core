//go:build !linux && !darwin

package qbittorrent

import "os"

// symlinkFreeIdentity has no single-call symlink-free open here, so pinRoot
// falls back to the component walk.
func symlinkFreeIdentity(string) (os.FileInfo, error) {
	return nil, errNoSymlinkFreeOpen
}
