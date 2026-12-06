//go:build !windows

package store

import "os"

// publishPrivateFile atomically installs a file whose contents have already
// been fsynced. The caller follows it with syncPublishedDirectory so the new
// name is durable as well.
func publishPrivateFile(source, destination string) error {
	return os.Rename(source, destination)
}

// syncPublishedDirectory is the POSIX rename durability barrier.
func syncPublishedDirectory(path string) error {
	return syncDir(path)
}
