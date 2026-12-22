//go:build !windows

package libencrypt

import (
	"os"
	"path/filepath"
)

func publishStagedFile(source, destination string) error {
	return os.Rename(source, destination) // #nosec G703 -- sibling temporary file in the library layout
}

func syncPublishedFile(path string) error {
	return syncDirs([]string{filepath.Dir(path)})
}
