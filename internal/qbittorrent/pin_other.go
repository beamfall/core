//go:build !linux && !darwin

package qbittorrent

import "os"

// symlinkFreeOpen has no single-call symlink-free open here, so pinRoot
// falls back to the component walk.
func symlinkFreeOpen(string) (*os.File, error) {
	return nil, errNoSymlinkFreeOpen
}
