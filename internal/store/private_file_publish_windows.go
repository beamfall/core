//go:build windows

package store

import "golang.org/x/sys/windows"

// publishPrivateFile installs an fsynced private file and asks Windows not to
// return until the move has been flushed to disk. Go opens directories with
// read access, while FlushFileBuffers requires a writable handle, so the POSIX
// directory-fsync sequence is not available through os.File.Sync on Windows.
// MOVEFILE_WRITE_THROUGH is the strongest supported same-volume publication
// barrier and avoids turning a successful rollback copy into an access-denied
// migration failure solely because a directory handle cannot be flushed.
func publishPrivateFile(source, destination string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// syncPublishedDirectory is a no-op because publishPrivateFile's write-through
// move is the Windows durability barrier. Attempting os.File.Sync on the
// read-only directory handle would fail even after a successful publication.
func syncPublishedDirectory(string) error {
	return nil
}
