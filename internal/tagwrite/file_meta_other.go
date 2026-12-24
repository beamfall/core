//go:build !linux && !darwin

package tagwrite

import (
	"io/fs"
	"os"
)

func copyFileAttrs(_, _ *os.File) {}

func readAccessRules(*os.File) accessRules { return accessRules{} }

const rulesHoldMode = false

func setAccessRules(*os.File, accessRules) error { return nil }

func dropAccessRules(*os.File) {}

func (r accessRules) leastRights() fs.FileMode { return 0 }

func (r accessRules) forOtherGroup(fs.FileMode) accessRules { return r }
