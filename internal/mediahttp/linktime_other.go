//go:build !darwin && !linux

package mediahttp

import (
	"io/fs"
	"time"
)

// linkChangedAt cannot read a link's change time on this platform, so every
// link on a cataloged file's directory path fails closed.
func linkChangedAt(fs.FileInfo) (time.Time, bool) { return time.Time{}, false }
