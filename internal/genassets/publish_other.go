//go:build !unix

package genassets

import "io/fs"

type fileID struct {
	dev uint64
	ino uint64
}

func fileIdentity(fs.FileInfo) (fileID, bool) {
	return fileID{}, false
}
