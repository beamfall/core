//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
)

func createPrivateStagingFile(dir string) (*os.File, string, error) {
	tmp, err := os.CreateTemp(dir, ".encrypted-library-backup-*.tmp")
	if err != nil {
		return nil, "", err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		removePrivateStagingFile(name)
		return nil, "", err
	}
	info, err := tmp.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		_ = tmp.Close()
		removePrivateStagingFile(name)
		if err != nil {
			return nil, "", err
		}
		return nil, "", errors.New("private staging file permissions unavailable")
	}
	return tmp, name, nil
}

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
