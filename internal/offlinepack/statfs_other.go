//go:build !unix

package offlinepack

import "math"

// diskFreeBytes has no portable statfs here, so the free-space preflight
// admits the build; the storage quotas still apply.
func diskFreeBytes(string) (uint64, error) { return math.MaxUint64, nil }
