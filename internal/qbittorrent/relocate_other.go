//go:build !unix

package qbittorrent

// isCrossDevice cannot detect EXDEV on non-unix platforms, so a failed
// hardlink is always treated as a real failure rather than a copy trigger.
// Beamfall ships on darwin/linux (the unix build); this stub keeps the package
// buildable elsewhere.
func isCrossDevice(error) bool {
	return false
}

// sourceOpenFlags adds nothing elsewhere; the identity check after the open
// still refuses a swapped source.
const sourceOpenFlags = 0

// holdAdmittedOpen is false here: Go opens files on Windows without
// FILE_SHARE_DELETE, so a held handle would stop the hardlink staging name
// and the seed itself from being removed or renamed. The identity check then
// relies on the file ID plus the size and modification time (sameAdmitted).
const holdAdmittedOpen = false

func isNoFollowRefusal(error) bool {
	return false
}
