//go:build !windows

package lanorigin

import (
	"errors"
	"os"
)

func secureRootDirectory(root *os.Root, name string) error {
	if err := root.Chmod(name, 0o700); err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		return ErrStoreUnavailable
	}
	return nil
}

func secureRootFile(_ *os.Root, _ string, file *os.File) error {
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	return validatePrivateFile(file)
}

func validatePrivateFile(file *os.File) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return ErrStoreCorrupt
	}
	return nil
}

func publishRootFile(root *os.Root, source, destination string) error {
	return root.Rename(source, destination)
}

func syncRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	err = dir.Sync()
	return errors.Join(err, dir.Close())
}
