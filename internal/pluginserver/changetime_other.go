//go:build !linux && !darwin

package pluginserver

import (
	"os"
	"time"
)

// fileChangeTime is unknown here, so every request verifies the artifact.
func fileChangeTime(os.FileInfo) (time.Time, bool) { return time.Time{}, false }
