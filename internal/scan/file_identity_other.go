//go:build !darwin && !linux

package scan

import (
	"io/fs"

	"github.com/beamfall/core/internal/store"
)

// fileIdentityOf has no inode numbers to read here, so change detection falls
// back to size and mtime (CORE-0701).
func fileIdentityOf(fs.FileInfo) store.FileIdentity { return store.FileIdentity{} }
