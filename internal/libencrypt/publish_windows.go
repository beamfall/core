package libencrypt

import "golang.org/x/sys/windows"

// stagedAtomicWrite has already flushed the file. Windows cannot flush a
// read-only directory handle, so make the same-directory rename write through.
func publishStagedFile(source, destination string) error {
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

// The write-through move is the publication barrier on Windows.
func syncPublishedFile(string) error { return nil }
