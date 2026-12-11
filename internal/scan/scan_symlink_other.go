//go:build !unix

package scan

import "io/fs"

func identityOf(fs.FileInfo) (dirIdentity, bool) {
	return dirIdentity{}, false
}
