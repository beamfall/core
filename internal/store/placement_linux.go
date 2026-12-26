//go:build linux

package store

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameMediaUploadNoReplace(fd int, from, to string) error {
	return unix.Renameat2(fd, from, fd, to, unix.RENAME_NOREPLACE)
}

func platformDataDirFilesystem(dataDir string) (dataDirFilesystem, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return dataDirFilesystem{}, err
	}
	return filesystemAt(dataDir)
}

// filesystemAt describes the file system that holds path, which must exist.
func filesystemAt(path string) (dataDirFilesystem, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return dataDirFilesystem{}, err
	}
	return classifyDataDirFilesystem("", int64(stat.Type)), nil
}
