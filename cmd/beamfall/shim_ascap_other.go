//go:build unix && !linux

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// execUnderAddressSpaceCap lowers RLIMIT_AS to want and replaces this process
// with path. Only Linux charges the runtime's reservations against the cap
// (see the Linux version), so here the plain sequence is safe.
func execUnderAddressSpaceCap(path string, argv, env []string, want uint64) error {
	if err := capRlimit(unix.RLIMIT_AS, want); err != nil && !errors.Is(err, unix.EINVAL) {
		return fmt.Errorf("lowering RLIMIT_AS: %w", err)
	}
	return replaceProcess(path, argv, env)
}
