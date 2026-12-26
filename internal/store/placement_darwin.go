//go:build darwin

package store

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameMediaUploadNoReplace(fd int, from, to string) error {
	return unix.RenameatxNp(fd, from, fd, to, unix.RENAME_EXCL)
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
	return classifyDataDirFilesystem(fsTypeName(stat.Fstypename[:]), 0), nil
}

func fsTypeName(raw []byte) string {
	out := make([]byte, 0, len(raw))
	for _, c := range raw {
		if c == 0 {
			break
		}
		out = append(out, c)
	}
	return string(out)
}
