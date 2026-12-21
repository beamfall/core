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

func isNoFollowRefusal(error) bool {
	return false
}
