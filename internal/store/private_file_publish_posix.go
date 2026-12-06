//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
)

// publishPrivateFile atomically installs a file whose contents have already
// been fsynced. The caller follows it with syncPublishedDirectory so the new
// name is durable as well.
func publishPrivateFile(source, destination string) error {
	dir := filepath.Clean(filepath.Dir(destination))
	if filepath.Clean(filepath.Dir(source)) != dir {
		return errors.New("private file publication requires one directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(source), filepath.Base(destination))
}

// syncPublishedDirectory is the POSIX rename durability barrier.
func syncPublishedDirectory(path string) error {
	return syncDir(path)
}
