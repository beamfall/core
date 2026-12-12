//go:build windows

package app

import "os"

// sameDevice has no volume identity from os.FileInfo on Windows, so callers
// fall back to the path-containment check. Volume-serial identity is open on
// CORE-1042.
func sameDevice(_, _ os.FileInfo) (same, ok bool) { return false, false }
